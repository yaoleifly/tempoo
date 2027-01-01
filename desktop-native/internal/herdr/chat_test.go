package herdr

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

const testPermission = `╭──────────────────────────────────────────────────────────╮
│ Bash command                                             │
│                                                          │
│   rm -rf build                                           │
│   Remove the build folder                                │
│                                                          │
│ Do you want to proceed?                                  │
│ ❯ 1. Yes                                                 │
│   2. Yes, and don't ask again for rm commands in ~/x     │
│   3. No, and tell Claude what to do differently (esc)    │
╰──────────────────────────────────────────────────────────╯`

func mustPrompt(t *testing.T, s string) *PendingPrompt {
	t.Helper()
	p := ParsePrompt(s)
	if p == nil {
		t.Fatalf("no prompt in %q", s)
	}
	return p
}

func TestParsePrompt(t *testing.T) {
	p := mustPrompt(t, testPermission)
	if *p.Question != "Do you want to proceed?" || len(p.Options) != 3 || p.Cursor != 0 || p.Submit != nil {
		t.Fatalf("permission: %+v", p)
	}
	if p.Options[1].Label != "Yes, and don't ask again for rm commands in ~/x" {
		t.Fatal(p.Options[1].Label)
	}
	if n, _ := p.StepsTo(p.RowOfOption(2)); n != 2 {
		t.Fatal(n)
	}
	if p.Context == nil || p.Context.Title != "Bash command" || *p.Context.Command != "rm -rf build" || !reflect.DeepEqual(p.Context.Detail, []string{"Remove the build folder"}) {
		t.Fatalf("context %+v", p.Context)
	}
	side := "✻ Waiting for 5 background agents to finish\n\n──────────────────────────────────────────────────────────────│staged.\n Bash command · from the fork agent                           │Run `git add`\n Clone plugins repo and fetch PR heads                        │see counts.\n╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌│\n │ cd ~/magpie-wt/ && git clone -q https://github.com/a/plug    │───────────\n │ plugins-rr && git log --oneline -1                           │ 167      }\n╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌│ 168   return\n │ Dangerous rm operation not ruled out                         │ 169    }\n\n Do you want to proceed?                                      │ 170 -  var\n ❯ 1. Yes                                                     │ 170 +  var\n   2. No                                                      │     +IP\n\n Esc to cancel · Tab to amend                                 │"
	p = mustPrompt(t, side)
	if *p.Question != "Do you want to proceed?" || p.Context == nil || p.Context.Title != "Bash command · from the fork agent" ||
		*p.Context.Command != "cd ~/magpie-wt/ && git clone -q https://github.com/a/plug plugins-rr && git log --oneline -1" ||
		!reflect.DeepEqual(p.Context.Notes, []string{"Dangerous rm operation not ruled out"}) {
		t.Fatalf("side: %+v %+v", p, p.Context)
	}
	if mustPrompt(t, "Pick one\n❯ 1. Red\n  2. Blue").Context != nil {
		t.Fatal("context without panel")
	}
	p = mustPrompt(t, strings.Replace(strings.Replace(testPermission, "❯ 1. Yes ", "  1. Yes ", 1), "  3. No,", "❯ 3. No,", 1))
	if p.Cursor != 2 || !reflect.DeepEqual(MoveKeys(-2), []string{"up", "up"}) {
		t.Fatal(p.Cursor)
	}
	p = mustPrompt(t, " ☐ Features\nWhich features should ship?\n❯ 1. [ ] Search\n  2. [✔] Sync\n  3. [ ] Type something\n  Submit")
	if p.Submit == nil || p.Submit.Row != 3 || !p.IsFreeText(2) || p.IsFreeText(0) || *p.Options[1].Checked != true {
		t.Fatalf("multi %+v", p)
	}
	// A changes panel beside the question runs into the Submit row.
	p = mustPrompt(t, "Which can go?\n  1. [ ] Mine                                                         New file not yet staged.\n❯ 2. [✔] Runs                                                         ───────────────────\n  3. [ ] Type something                                               bun (untracked)\n     Submit                                                           ───────────────────\n──────────────────────────────────────────────────────────────────── ───────────────────\n  5. Chat about this                                                  New file not yet staged.")
	if p.Submit == nil || p.Submit.Row != 3 || p.Cursor != 1 {
		t.Fatalf("submit beside a panel %+v", p)
	}
	p = mustPrompt(t, "Edit file                         │ src/a.ts\n                                  │ - let a = 1\nDo you want to make this edit?    │ + let a = 2\n❯ 1. Yes                          │\n  2. Yes, allow all edits         │ 3. not an option\n  3. No                           │")
	if *p.Question != "Do you want to make this edit?" || p.Options[2].Label != "No" {
		t.Fatalf("panel %+v", p.Options)
	}
	if ParsePrompt("$ ls\nREADME.md\n1. only one item") != nil {
		t.Fatal("plain")
	}
	a := mustPrompt(t, testPermission)
	b := mustPrompt(t, strings.Replace(strings.Replace(testPermission, "❯ 1. Yes ", "  1. Yes ", 1), "  2. Yes,", "❯ 2. Yes,", 1))
	if !IsSameQuestion(a, b) || IsSameQuestion(a, mustPrompt(t, strings.Replace(testPermission, "rm commands", "git commands", 1))) {
		t.Fatal("same question")
	}
}

func TestModels(t *testing.T) {
	eq := func(got, want any) {
		t.Helper()
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %#v want %#v", got, want)
		}
	}
	eq(ImagePathsIn("- 全开：/private/tmp/a-b/wide-top.png\n- 半开：/tmp/book.png。"), []string{"/private/tmp/a-b/wide-top.png", "/tmp/book.png"})
	eq(ImagePathsIn("截图在 `/tmp/a.png`，和 ~/Desktop/b.JPG"), []string{"/tmp/a.png", "~/Desktop/b.JPG"})
	eq(ImagePathsIn("(/tmp/x.webp)"), []string{"/tmp/x.webp"})
	eq(ImagePathsIn("https://example.com/a.png and src/b.png and /tmp/a.png.bak and /tmp/notes.txt"), []string(nil))
	// Windows: a drive starts a path, either slash (Discord: czr).
	eq(ImagePathsIn(`见 C:\Users\zoe\shot.png，和 D:/pics/a.JPG`), []string{`C:\Users\zoe\shot.png`, "D:/pics/a.JPG"})
	eq(ImagePathsIn(`abC:\x.png \\srv\a.png`), []string(nil))
	ups, rest := UploadImagesIn(`C:\Users\zoe\AppData\Roaming\alma\herdr\uploads\20261207-103908-872fed8d.png 那你在alma看看`)
	eq(ups, []string{`C:\Users\zoe\AppData\Roaming\alma\herdr\uploads\20261207-103908-872fed8d.png`})
	eq(rest, "那你在alma看看")
	ups, rest = UploadImagesIn(`"/Users/y/Library/Application Support/alma/herdr/uploads/a.png" /Users/y/Library/x/herdr/uploads/20261207-1/b c.JPG.png look`)
	eq(ups, []string{"/Users/y/Library/Application Support/alma/herdr/uploads/a.png"})
	eq(rest, "/Users/y/Library/x/herdr/uploads/20261207-1/b c.JPG.png look")
	ups, rest = UploadImagesIn("/tmp/a.png and herdr/uploads/x.pdf")
	eq(len(ups), 0)
	eq(rest, "/tmp/a.png and herdr/uploads/x.pdf")
	ev := ParseNoticeEvent(`Background command "Run e2e for the fixes on mac1" completed (exit code 0)`)
	eq([]string{ev.Subject, ev.Name, ev.State}, []string{"command", "Run e2e for the fixes on mac1", "done"})
	eq(ParseNoticeEvent(`Background command "vet" failed with exit code 2`).State, "failed")
	eq(ParseNoticeEvent(`Agent "w38 launch reveal + palette" is waiting on its own background work`).State, "waiting")
	eq(ParseNoticeEvent(`Agent "w40" was stopped`).State, "stopped")
	m := ParseNoticeEvent(`Monitor "deploy" fired: build green`)
	eq([]string{m.Subject, m.State, m.Rest}, []string{"monitor", "other", "fired: build green"})
	bt := ParseNoticeEvent(`Background task "Send real-time Discord ack replies" failed`)
	eq([]string{bt.Subject, bt.Name, bt.State}, []string{"task", "Send real-time Discord ack replies", "failed"})
	eq(ParseNoticeEvent("Agent \"a\" finished\nand more") == nil, true)
	it, ok := ParseChatItem(map[string]any{
		"id": "ev1", "kind": "notice", "time": "2026-12-16T10:02:31.859Z", "text": `Agent "Wave1Systemd" finished`,
		"tool": map[string]any{"id": "Wave1Systemd", "name": "Agent", "done": true, "started_at": "2026-12-16T09:35:34.714Z", "result": "### OK"},
	})
	eq(ok && it.Tool != nil && !it.Tool.StartedAt.IsZero(), true)
	eq(it.Time.Sub(it.Tool.StartedAt).Round(time.Second).String(), "26m57s")
	eq(ModelDisplayName("claude-opus-5-5"), "Opus 5.5")
	eq(ModelDisplayName("claude-haiku-4-5-20251001"), "Haiku 4.5")
	eq(ModelDisplayName("claude-opus-4-20250514"), "Opus 4")
	eq(ModelDisplayName("claude-sonnet-5-5[1m]"), "Sonnet 5.5 (1M)")
	eq(ModelDisplayName("gpt-6-astra"), "gpt-6-astra")
	eq(ModelDisplayName("opus"), "Opus")
	eq(ModelDisplayName("Sonnet[1m]"), "Sonnet (1M)")
	cut := TruncateMiddle("~/workspace/projects/some/deeply/nested/folder/alma", 24)
	eq(len([]rune(cut)), 24)
	eq(strings.HasSuffix(cut, "folder/alma") && strings.HasPrefix(cut, "~/work"), true)
	eq([]string{CompactTokens(950), CompactTokens(1000), CompactTokens(1234), CompactTokens(135280), CompactTokens(1_200_000)}, []string{"950", "1k", "1.2k", "135k", "1.2M"})
	eq(ClaudeSuggestion("some output\r\n────\r\n❯ \x1b[2mrun the tests\x1b[0m\r\n────\r\n"), "run the tests")
	eq(ClaudeSuggestion("❯ hello there\r\n"), "")
	// Herdr Core's repaint: "\x1b[0;2m" for dim (real line from hc 0.1.16).
	eq(ClaudeSuggestion("────\n❯ \x1b[0;2m继续\x1b[0m\n────"), "继续")
	eq(*AgentStatusLineOf("❯ B这界面是啥?\n\n✳ Compacting conversation… (40s · ↓ 2.6k tokens)\n\n────────\n❯ \n────────\n  Opus 5.5 │ magpie (main*)\n"), StatusLine{"Compacting conversation…", 40_000, true})
	eq(*AgentStatusLineOf("· Beaming… (3m 12s · ↓ 911 tok     │6 files changed\n  ⎿  Tip: run /remote-control       │x\n\n─────────│────\n❯               │…builder.yml"), StatusLine{"Beaming…", 192_000, true})
	// Box drawing sharing the spinner row (366e3475).
	eq(*AgentStatusLineOf("✻ Onioning… (22s · ↓ 767 tokens)      ╭──────────\n\n────\n❯ \n────"), StatusLine{"Onioning…", 22_000, true})
	eq(*AgentStatusLineOf("✻ Onioning… (22s · ↓ 767 tokens) ────────\n\n────\n❯ \n────"), StatusLine{"Onioning…", 22_000, true})
	eq(*AgentStatusLineOf("Next scan.\r\n\r\n* Waiting for 3 background agents to finish\r\n\r\n────\r\n❯ 继续\r\n────"), StatusLine{"Waiting for 3 background agents to finish", -1, false})
	eq(AgentStatusLineOf("• Ran ls\n\n• Working (12s • esc to interrupt)\n\n› Ask Codex").Text, "Working")
	eq(AgentStatusLineOf("• Ran ls\n\n› Ask Codex") == nil, true)
	eq(AgentStatusLineOf("✻ Sautéed for 2s · done 11:01 PM\n\n────\n❯ \n────").Live, false)
	eq(AgentStatusLineOf("Done.\n\n────\n❯ \n────") == nil, true)
	// CodeBuddy: its own spinner, its tip and a waiting message above a >
	// between two rules (X: @0xKafki). A quoted line is no input box.
	cbFoot := "\n────────\n>\n────────\nfake-1 · ← for agents · ? for shortcuts"
	eq(*AgentStatusLineOf("✹ Waking… (4s · streaming · ↓ 2 tokens)\n  └ Tip: Drag & drop a file into the box to attach it.\n Messages to be submitted after next tool call (press esc to interrupt and send immediately)\n ↳ queued words" + cbFoot), StatusLine{"Waking…", 4_000, true})
	eq(AgentStatusLineOf("✔ Worked for 1s\n"+cbFoot) == nil, true)
	eq(AgentStatusLineOf("✹ Waking… (4s · streaming)\n\n> quoted words") == nil, true)
	// omp working rows above its `band` composer (`╰─`) and child job line (`└─`).
	eq(*AgentStatusLineOf("  ⎋ Inspect CreateTweet Relay mutation                                   🐦 TWEETS: Monitor\n  └─ ⟳ Send replies ▸ [2/18]                                             3m18s\n ⠇ 8h > ◕ Gemini 4 Neon > 📁 ~/magpie > 16%\n╰─"), StatusLine{"Inspect CreateTweet Relay mutation", -1, true})
	eq(*AgentStatusLineOf("  Esc Reading agy-tui/index.mjs lines 1-80                 💳 PLAN\n ⠦ 8h > ◕ Gemini 4 Neon\n╰─"), StatusLine{"Reading agy-tui/index.mjs lines 1-80", -1, true})
	eq(*AgentStatusLineOf(" ⠋ Compacting context… (Esc to cancel)\n ⠦ 8h > ◕ Gemini 4 Neon\n╰─"), StatusLine{"Compacting context…", -1, true})
	eq(AgentStatusLineOf("  Esc to cancel\n ⠦ 8h > ◕ Gemini 4 Neon\n╰─") == nil, true)
	eq(AgentStatusLineOf("                                           💬 DISC: Redesign side-panel\n π > ◕ Gemini 4 Neon > 📁 ~/alma > 27%\n╰─") == nil, true)
	q, ok := SlashQuery("/skill:br")
	eq([]any{q, ok}, []any{"skill:br", true})
	_, ok = SlashQuery("/Users/me/shot.png")
	eq(ok, false)
	mq, at, ok := MentionQuery("use $rev")
	eq([]any{mq, at, ok}, []any{"rev", 4, true})
	mq, at, ok = MentionQuery("$")
	eq([]any{mq, at, ok}, []any{"", 0, true})
	_, _, ok = MentionQuery("costs $5 now")
	eq(ok, false)
	_, _, ok = MentionQuery("echo a$b")
	eq(ok, false)
}

// Claude Code's "@" list: its subagents (X: @Michael25651150).
func TestAgentMentions(t *testing.T) {
	eq := func(got, want any) {
		t.Helper()
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %#v, want %#v", got, want)
		}
	}
	eq([]string{MentionSigil("claude"), MentionSigil("codex"), MentionSigil("pi")}, []string{"@", "$", ""})
	mq, at, ok := MentionQueryOf("@", "ask @code")
	eq([]any{mq, at, ok}, []any{"code", 4, true})
	mq, at, ok = MentionQueryOf("@", "@")
	eq([]any{mq, at, ok}, []any{"", 0, true})
	mq, _, ok = MentionQueryOf("@", "@agent-tools:te")
	eq([]any{mq, ok}, []any{"agent-tools:te", true})
	_, _, ok = MentionQueryOf("@", "mail me@example")
	eq(ok, false)
	_, _, ok = MentionQueryOf("@", "@code-reviewer look")
	eq(ok, false)
	_, _, ok = MentionQueryOf("$", "@x")
	eq(ok, false)
	_, _, ok = MentionQueryOf("/", "/x")
	eq(ok, false)
	list := []SlashCommand{
		{Name: "code-reviewer", Description: "Reviews code", Source: "agent"},
		{Name: "tools:tester", Description: "Writes tests for the code", Source: "agent"},
		{Name: "Explore", Description: "Explores a codebase", Source: "agent"},
	}
	names := func(l []SlashCommand) []string {
		out := []string{}
		for _, c := range l {
			out = append(out, c.Name)
		}
		return out
	}
	eq(names(MatchMentions("@", list, "")), []string{"code-reviewer", "tools:tester", "Explore"})
	eq(names(MatchMentions("@", list, "te")), []string{"tools:tester"})
	eq(names(MatchMentions("@", list, "agent-exp")), []string{"Explore"})
	eq(names(MatchMentions("@", list, "AGENT-")), []string{"code-reviewer", "tools:tester", "Explore"})
	// A description is no match for "@": "@code" lists the reviewer only.
	eq(names(MatchMentions("@", list, "code")), []string{"code-reviewer"})
	// codex's "$" list matches descriptions too, as before.
	eq(names(MatchMentions("$", list, "code")), []string{"code-reviewer", "tools:tester", "Explore"})
	eq(MentionText("@", "tools:tester"), "@agent-tools:tester")
	eq(MentionText("$", "deploy"), "$deploy")
}

func TestSupersededNotices(t *testing.T) {
	n := func(id, text string) ChatItem { return ChatItem{ID: id, Kind: KindNotice, Text: text} }
	items := []ChatItem{
		n("w1", `Agent "chunk 1" is waiting on its own background work`),
		{ID: "a1", Kind: KindAssistant, Text: "Still waiting."},
		n("w2", `Agent "chunk 1" is waiting on its own background work`),
		n("o1", `Agent "chunk 2" is waiting on its own background work`),
		n("w3", `Agent "chunk 1" is waiting on its own background work`),
		n("c1", `Background command "chunk 1" completed (exit code 0)`),
		n("d1", `Agent "chunk 3" finished`),
		n("d2", `Agent "chunk 3" finished`),
	}
	got := SupersededNotices(items)
	want := map[string]bool{"w1": true, "w2": true}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for id := range want {
		if !got[id] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
	if SupersededNotices(items[:1]) != nil {
		t.Fatal("a lone notice is hidden")
	}
}
