package herdr

import (
	"strings"
	"testing"
)

// Claude Code's "Teach auto mode" dialog, as the screen showed it to
// melvin0713_nnm (Discord): no numbers, fields with values, and Continue.
const teachAutoModeScreen = `  要接 #611 的话我现在就开始 ff 分支 + 重跑检查集；想先看 #634/#632 的提案内容也可以，你说。

✻ Cogitated for 5m 24s · done 20:01
────────────────────────────────────────────────────────────────────────────────
  ───────────────────────
  Teach auto mode about your environment?

  Claude Code reads this project, your recent Claude sessions, and optionally your shell history and other
  repositories. Claude analyzes this data and customizes auto mode to make better decisions.

  ❯ How you use Claude here     ‹ Mixed ›
    Also scan shell history     true
    Also scan your other repos  false

    Continue

  ←/→ to change · Enter to continue · Esc to cancel
`

func TestParsePromptBareDialog(t *testing.T) {
	if !ScreenDialog(teachAutoModeScreen) {
		t.Fatal("ScreenDialog: the hints under the dialog were not seen")
	}
	p := ParsePrompt(teachAutoModeScreen)
	if p == nil {
		t.Fatal("no prompt")
	}
	if !p.Bare || !p.Cancel {
		t.Fatalf("Bare %v Cancel %v", p.Bare, p.Cancel)
	}
	if p.Question == nil || *p.Question != "Teach auto mode about your environment?" {
		t.Fatalf("question %v", p.Question)
	}
	if p.Context == nil || len(p.Context.Title) < 40 {
		t.Fatalf("context %+v", p.Context)
	}
	want := []PromptOption{
		{Label: "How you use Claude here", Value: "Mixed", Cycles: true, Selected: true},
		{Label: "Also scan shell history", Value: "true"},
		{Label: "Also scan your other repos", Value: "false"},
		{Label: "Continue"},
	}
	if len(p.Options) != len(want) {
		t.Fatalf("options %+v", p.Options)
	}
	for i, w := range want {
		o := p.Options[i]
		if o.Label != w.Label || o.Value != w.Value || o.Cycles != w.Cycles || o.Selected != w.Selected {
			t.Errorf("option %d = %+v, want %+v", i, o, w)
		}
	}
	if p.Cursor != 0 {
		t.Fatalf("cursor %d", p.Cursor)
	}
	if s, ok := p.StepsTo(p.RowOfOption(3)); !ok || s != 3 {
		t.Fatalf("steps to Continue = %d %v", s, ok)
	}
}

// pi's select list: an arrow on the row, the keys in lower case.
func TestParsePromptBarePi(t *testing.T) {
	screen := " Which database should I use?\n\n   → Postgres\n     SQLite\n     Let me type my own\n\n ↑↓ navigate • enter select • esc cancel\n"
	p := ParsePrompt(screen)
	if p == nil || len(p.Options) != 3 || p.Options[0].Label != "Postgres" || p.Cursor != 0 {
		t.Fatalf("%+v", p)
	}
	if p.Question == nil || *p.Question != "Which database should I use?" {
		t.Fatalf("question %v", p.Question)
	}
}

// An idle Claude Code: its composer's ❯ is no question.
func TestParsePromptBareIdle(t *testing.T) {
	screen := "⏺ Done.\n\n────────\n❯ Try \"refactor the parser\"\n────────\n  ? for shortcuts      ⏵⏵ auto mode on (shift+tab to cycle)\n"
	if ScreenDialog(screen) || ParsePrompt(screen) != nil {
		t.Fatal("an idle composer was taken for a question")
	}
	working := "✻ Thinking… (12s · esc to interrupt)\n────────\n❯ \n────────\n"
	if ScreenDialog(working) || ParsePrompt(working) != nil {
		t.Fatal("a working agent was taken for a question")
	}
}

// A numbered question is read as before.
func TestParsePromptNumberedUnchanged(t *testing.T) {
	screen := " Which one?\n\n ❯ 1. Red\n   2. Blue\n\n Enter to select · Esc to cancel\n"
	p := ParsePrompt(screen)
	if p == nil || p.Bare || len(p.Options) != 2 || p.Options[1].Label != "Blue" {
		t.Fatalf("%+v", p)
	}
}

// Antigravity (agy) at work: "esc to cancel" under its input box all through
// the turn, and the reply above it ending in a numbered list of suggestions.
// That list is no question (Discord, 2026-11-25: the suggestions stayed
// pinned over the composer after the next message).
func TestScreenDialogAgyWorking(t *testing.T) {
	rule := strings.Repeat("─", 60)
	reply := []string{
		"      ▄▀▀▄        Antigravity CLI 1.5.10",
		rule,
		"> 继续",
		"  六、当下最务实的 4 条行动建议",
		"  1. 先把 CI 跑绿",
		"  2. 补上回归测试",
		"  3. 拆分大文件",
		"  4. 更新文档",
		"",
	}
	working := append(append([]string{}, reply...), "⠋ Thinking...", rule, ">", rule, "esc to cancel                       auto · Gemini 3.8 Flash · high")
	if ScreenDialog(strings.Join(working, "\n")) {
		t.Fatal("agy's working footer was taken for a dialog's keys")
	}
	// The footer on the box's bottom edge.
	joined := append(append([]string{}, reply...), "⠋ Thinking...", rule, "> ", rule+" esc to cancel")
	if ScreenDialog(strings.Join(joined, "\n")) {
		t.Fatal("agy's footer on the box's edge was taken for a dialog's keys")
	}
	// A hint in a status line's brackets.
	status := append(append([]string{}, reply...), "⠋ Thinking... (Enter/Esc to cancel)", rule, ">", rule, "? for shortcuts")
	if ScreenDialog(strings.Join(status, "\n")) {
		t.Fatal("a status line's hint was taken for a dialog's keys")
	}
	// Idle: the reply's list is no question either.
	idle := append(append([]string{}, reply...), rule, ">", rule, "? for shortcuts")
	if ScreenDialog(strings.Join(idle, "\n")) {
		t.Fatal("an idle agy was taken for a dialog")
	}
}

// agy at work under herdr's "blocked" (X: @Orz_C): the message sent last
// and the lines printed after it are no list to pick from.
func TestParsePromptAgyWorkingSentMessage(t *testing.T) {
	rule := strings.Repeat("─", 60)
	talk := []string{
		"> 测试12345， 忽略这条消息",
		"  ● [09:07:48] cron (28 */2 * * *) running",
		"  ● [09:07:48] cron (every 30 minutes) running",
		"",
		"⣿ Working...",
	}
	for _, tail := range [][]string{
		{rule, ">", rule, "esc to cancel                       auto · Gemini 4 Neon · high"},
		{rule, "> ", rule + " esc to cancel"},
	} {
		if p := ParsePrompt(strings.Join(append(append([]string{}, talk...), tail...), "\n")); p != nil {
			t.Fatalf("read a question off agy at work: %+v", p)
		}
	}
	// A dialog in the input box's place is still read.
	dialog := append(append([]string{}, talk[:3]...), rule, " Allow this?", " → Yes", "   No", "", " enter select · esc cancel")
	if p := ParsePrompt(strings.Join(dialog, "\n")); p == nil || len(p.Options) != 2 {
		t.Fatalf("dialog: %+v", p)
	}
}

// agy at work shows its input box, which no dialog leaves up; its pickers
// take the box's place.
func TestInputBoxShowsAgy(t *testing.T) {
	rule := strings.Repeat("─", 60)
	working := strings.Join([]string{"> 测试12345， 忽略这条消息", "", "⣿ Working...", rule, ">", rule, "esc to cancel     auto · Gemini 4 Neon · high"}, "\n")
	if !InputBoxShows(working) {
		t.Fatal("agy at work: input box not seen")
	}
	if !InputBoxShows(strings.Join([]string{"⣿ Working...", rule, "> ", rule + " esc to cancel"}, "\n")) {
		t.Fatal("agy at work, keys on the box's edge: input box not seen")
	}
	if InputBoxShows(agyModelScreen) {
		t.Fatal("agy's /model picker read as its input box")
	}
	if InputBoxShows(" Allow this?\n → Yes\n   No\n\n enter select · esc cancel") {
		t.Fatal("a dialog read as an input box")
	}
	if InputBoxShows(strings.Join([]string{rule, ">", rule}, "\n")) {
		t.Fatal("no keys under it: nothing to tell")
	}
}

// A numbered question whose keys offer Esc can be dismissed from the banner.
func TestParsePromptNumberedCancel(t *testing.T) {
	p := ParsePrompt(" Which one?\n\n ❯ 1. Red\n   2. Blue\n\n Enter to select · Esc to cancel\n")
	if p == nil || !p.Cancel {
		t.Fatalf("Esc to cancel: %+v", p)
	}
	p = ParsePrompt(" Do you want to proceed?\n ❯ 1. Yes\n   2. No\n")
	if p == nil || p.Cancel {
		t.Fatalf("no Esc offered: %+v", p)
	}
}

// agy 1.5.22's /model picker: the models with a cursor, a note on the
// current one, and the Effort slider that ←/→ move from any row (tovelo,
// Discord: the herdr tab had no way to set it).
const agyModelScreen = `────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
>
────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
Switch Model
  Search:
          ────────────────────
> Gemini 4 Neon     (current)
  Gemini 4 Carbon
  Gemini 4 Hydrogen
  Orchestrator
  Claude Opus 5.5
  Claude Sonnet 5.5
  Effort  ◂      ●━━━━━━━━━━●━━━━━━━━━━◉──────────○      ▸
                low      medium      high       xhigh
            Deeper reasoning for complex problems — slower but stronger
Keyboard: ↑/↓ Navigate  ←/→ Effort  enter Select  esc Go Back
                                                                                             auto · Gemini 4 Neon · high
`

func TestParsePromptBareAgyEffort(t *testing.T) {
	if !ScreenDialog(agyModelScreen) {
		t.Fatal("ScreenDialog: agy's picker was not seen")
	}
	p := ParsePrompt(agyModelScreen)
	if p == nil {
		t.Fatal("no prompt")
	}
	if len(p.Options) != 7 {
		t.Fatalf("options %+v", p.Options)
	}
	if o := p.Options[0]; o.Label != "Gemini 4 Neon (current)" || o.Value != "" || o.Cycles || !o.Selected {
		t.Fatalf("current model %+v", o)
	}
	if o := p.Options[6]; o.Label != "Effort" || o.Value != "high" || !o.Cycles || !o.Free {
		t.Fatalf("effort %+v", o)
	}
	// Three stops, no xhigh, ◉ on the last.
	three := strings.Replace(agyModelScreen, "◂      ●━━━━━━━━━━●━━━━━━━━━━◉──────────○      ▸", "◂        ●━━━━━━━━━━━━━━●━━━━━━━━━━━━━━◉        ▸", 1)
	three = strings.Replace(three, "low      medium      high       xhigh", "  low          medium          high", 1)
	if p := ParsePrompt(three); p == nil || p.Options[6].Value != "high" {
		t.Fatalf("three stops %+v", p)
	}
	if got := sliderLevel("  Effort  ◂ ◉──○──○ ▸", []string{"x"}, 0, 1); got != "1/3" {
		t.Fatalf("no names = %q", got)
	}
}

// agy 1.5.25 as captured at work: its background tasks in a panel between
// the input box and the footer, and a queued message's footer with no keys
// in it. Both are the input box, not a question (X: @Orz_C, cron tasks
// running).
func TestInputBoxShowsAgyTasksAndQueue(t *testing.T) {
	rule := strings.Repeat("─", 120)
	model := "                                                           auto · Gemini 4 Neon · high · 1 task(s) · /tasks"
	head := []string{
		"> 用 shell 运行 sleep 40，然后回复 done",
		"",
		"● Running (sleep 40) (ctrl+o to expand)",
		"⣷  Running command... 8s",
	}
	tasks := append(append([]string{}, head...), "⢿  Loading...", rule, ">", rule,
		"  ● [22:47:17] sleep 40 running", "  ● [09:07:48] cron (every 30 minutes) running", rule, "esc to cancel"+model)
	if !InputBoxShows(strings.Join(tasks, "\n")) {
		t.Fatal("agy with a task panel: input box not seen")
	}
	if ScreenDialog(strings.Join(tasks, "\n")) {
		t.Fatal("agy's task panel read as a dialog")
	}
	idle := append(append([]string{}, head...), rule, ">", rule, "  ● [22:47:17] sleep 40 running", rule, "? for shortcuts"+model)
	if !InputBoxShows(strings.Join(idle, "\n")) {
		t.Fatal("agy idle with a task panel: input box not seen")
	}
	queued := append(append([]string{}, head...), "▸ 测试12345，忽略这条消息 (alt+m to send immediately)", rule, ">", rule,
		"  Press up to edit queued messages                                                           auto · Gemini 4 Neon · high")
	if !InputBoxShows(strings.Join(queued, "\n")) {
		t.Fatal("agy with a queued message: input box not seen")
	}
	// A dialog in the box's place over the task panel is still a dialog.
	dialog := append(append([]string{}, head...), rule, " Allow this?", " → Yes", "   No", rule, "  ● [22:47:17] sleep 40 running", rule, " enter select · esc cancel")
	if InputBoxShows(strings.Join(dialog, "\n")) {
		t.Fatal("a dialog over the task panel read as the input box")
	}
	// The trust dialog says the model too, and has no box.
	trust := "Do you trust the contents of this project?\n\n> Yes, I trust this folder\n  No, exit\n\n  ↑/↓ Navigate · enter Confirm\n" + model
	if InputBoxShows(trust) {
		t.Fatal("agy's trust dialog read as the input box")
	}
}

// agy with active subagents / swarm rows under its input box while working:
// the wrapped user message above the input box ("> 选A…\n  一定的…") must never
// be parsed as a bare choice menu ("Waiting for you").
func TestParsePromptAgySubagentsAndSwarmUnderInputBox(t *testing.T) {
	rule := strings.Repeat("─", 100)
	head := []string{
		strings.Repeat("─", 60),
		"> 选A，但是你要调整一下。首先，整个场景的质感还是没有像那个原推中那个视频的质感。其次，一定要有一定的",
		"  一定的动感在的，比如说他抽完烟进入进入汽车，然后发动汽车把车开走。",
		"",
		"○ Thought for 3m 9s",
		"● Calling 1 MCP tool (magpie/magpie-image__generation_result) (ctrl+o to expand)",
		"⣻ Calling MCP tool... 3s",
	}
	subagents := append(append([]string{}, head...),
		rule, ">", rule,
		"  ● Agent(image-generator: Keyframe Artist)  Working · 1m06s",
		"  ● Agent(self: Reviewer)  Running command · 42s",
		rule,
		"esc to cancel                                     accept-edits · Gemini Neon · xhigh · 2 subagents · /agents",
	)
	s := strings.Join(subagents, "\n")
	if !InputBoxShows(s) {
		t.Fatal("agy with subagents panel: input box not seen")
	}
	if ScreenDialog(s) {
		t.Fatal("agy with subagents panel read as a dialog")
	}
	if p := ParsePrompt(s); p != nil {
		t.Fatalf("agy with subagents panel parsed as prompt: %+v", p)
	}

	swarm := append(append([]string{}, head...),
		rule, ">", rule,
		"  ● Swarm(Perfect Shareable Artifact Cards (P0-P2))  coordinator: @desktop-ui … · 9 posts · alt+s board · alt+x dismiss",
		"  ● Agent(worker: Swarm Worker (android-ui))  Running command · 9m49s",
		"  ● Agent(worker: Swarm Worker (ios-ui))  Run xcodegen · 9m51s",
		"  ● Agent(worker: Swarm Worker (desktop-ui))  Running command · 9m53s",
		"  ● Agent(worker: Swarm Worker (backend))  Running command · 9m55s",
		"  ↓ 1 more",
		rule,
		"esc to cancel                                     accept-edits · Gemini Neon · xhigh · 5 subagents · /agents",
	)
	sw := strings.Join(swarm, "\n")
	if !InputBoxShows(sw) {
		t.Fatal("agy with swarm+overflow panel: input box not seen")
	}
	if ScreenDialog(sw) {
		t.Fatal("agy with swarm+overflow panel read as a dialog")
	}
	if p := ParsePrompt(sw); p != nil {
		t.Fatalf("agy with swarm+overflow panel parsed as prompt: %+v", p)
	}

	// Defense-in-depth: even with an unfamiliar panel under the input box,
	// a wrapped user message above the input box is never a bare menu.
	unknown := append(append([]string{}, head...),
		rule, ">", rule,
		"  Some future status panel line",
		rule,
		"esc to cancel                                     accept-edits · Gemini Neon · xhigh",
	)
	if p := ParsePrompt(strings.Join(unknown, "\n")); p != nil {
		t.Fatalf("wrapped message above input box parsed as prompt: %+v", p)
	}

	// A real dialog over a subagent panel is still recognized as a dialog.
	dialog := append(append([]string{}, head[:3]...),
		rule, " Allow this?", " → Yes", "   No",
		rule, "  ● Agent(self: Runner)  Working · 12s",
		rule, " enter select · esc cancel",
	)
	ds := strings.Join(dialog, "\n")
	if InputBoxShows(ds) {
		t.Fatal("dialog over subagent panel read as input box")
	}
	if !ScreenDialog(ds) {
		t.Fatal("dialog over subagent panel not read as dialog")
	}
	if p := ParsePrompt(ds); p == nil || len(p.Options) != 2 {
		t.Fatalf("dialog over subagent panel: %+v", p)
	}
}

// agy's quota dialog (testdata/agy-screens/quota-limit.txt): no numbers, a
// dim line under each choice that says what it does, level with the
// choices. Each line read as a choice of its own, six for three (yetone,
// 2026-12-18: the Chat view showed nothing).
func TestParsePromptBareAgyQuota(t *testing.T) {
	screen := agyScreen(t, "quota-limit.txt")
	if !ScreenDialog(screen) || InputBoxShows(screen) {
		t.Fatal("agy's quota dialog was not seen")
	}
	p := ParsePrompt(screen)
	if p == nil {
		t.Fatal("no prompt")
	}
	if p.Question == nil || *p.Question != "Quota limit reached  (Google AI Ultra)" {
		t.Fatalf("question %v", p.Question)
	}
	want := [][2]string{
		{"Add AI credits", "Purchase top-up credits in your browser"},
		{"Switch model", "Continue with another available model (/model)"},
		{"Not now", "Wait until quota resets Dec 21 at 9:39 PM"},
	}
	if len(p.Options) != len(want) {
		t.Fatalf("options %+v", p.Options)
	}
	for k, w := range want {
		if o := p.Options[k]; o.Label != w[0] || o.Detail != w[1] {
			t.Fatalf("option %d = %+v", k, o)
		}
	}
	if p.Cursor != 0 || !p.Options[0].Selected || !p.Cancel {
		t.Fatalf("cursor %d cancel %v", p.Cursor, p.Cancel)
	}
	// The cursor on the second choice: the same three.
	moved := strings.Replace(strings.Replace(screen, "> Add AI credits", "  Add AI credits", 1), "  Switch model", "> Switch model", 1)
	if p := ParsePrompt(moved); p == nil || len(p.Options) != 3 || p.Cursor != 1 {
		t.Fatalf("moved %+v", p)
	}
	// agy's model list under the same keys row keeps every row a choice.
	if p := ParsePrompt(agyModelScreen); p == nil || len(p.Options) != 7 || p.Options[1].Detail != "" {
		t.Fatalf("model list %+v", p)
	}
}
