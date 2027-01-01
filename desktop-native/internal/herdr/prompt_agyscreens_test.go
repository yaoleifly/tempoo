package herdr

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The screens in testdata/agy-screens are agy's (see its README); every
// client reads them the same way.

func agyScreen(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "agy-screens", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// X: @Orz_C, 2026-12-08: idle agy's answer ended in "1. … 2. …", herdr
// called the pane blocked, and the phone showed the two items as choices to
// pick.
func TestParsePromptAgyIdleNumberedList(t *testing.T) {
	for _, name := range []string{"report-2026-12-08-idle-list.txt", "idle-list.txt"} {
		s := agyScreen(t, name)
		if p := ParsePrompt(s); p != nil {
			t.Errorf("%s: read a prompt %q %+v, want none", name, derefStr(p.Question), p.Options)
		}
		if !InputBoxShows(s) {
			t.Errorf("%s: input box not seen", name)
		}
		if ScreenDialog(s) {
			t.Errorf("%s: read as a dialog", name)
		}
	}
}

func TestParsePromptAgyApprovalAndQuestion(t *testing.T) {
	p := ParsePrompt(agyScreen(t, "approval.txt"))
	if p == nil || derefStr(p.Question) != "Run this command?" || len(p.Options) != 4 || p.Cursor != 0 || p.Options[3].Label != "No, cancel" {
		t.Fatalf("approval: %+v", p)
	}
	q := ParsePrompt(agyScreen(t, "question.txt"))
	if q == nil || derefStr(q.Question) != "Question 1/1: Do you prefer red or blue?" || len(q.Options) != 3 || q.Cursor != 0 || q.Options[2].Label != "Write-in..." {
		t.Fatalf("question: %+v", q)
	}
	if q.IsFreeText(0) || q.IsFreeText(1) || !q.IsFreeText(2) || q.Options[2].WriteInOpen() || !q.Options[2].NoWordsYet() {
		t.Errorf("the write-in row: %+v", q.Options)
	}
	for _, name := range []string{"approval.txt", "question.txt"} {
		if InputBoxShows(agyScreen(t, name)) {
			t.Errorf("%s: input box seen in the dialog's place", name)
		}
	}
}

func TestParsePromptListAboveInputBox(t *testing.T) {
	// A message sent as a list sits under a rule with a ">" before it, like a cursor.
	sent := "> 1. fix the build\n  2. ship it\n\n● Done.\n\n────────────────────\n> \n────────────────────\n? for shortcuts\n"
	if p := ParsePrompt(sent); p != nil {
		t.Errorf("sent list read as a prompt: %+v", p.Options)
	}
	prose := "Steps:\n1. Build\n2. Test\n\nBoth pass on CI.\n› Write tests for @filename\n  ⏎ send\n"
	if p := ParsePrompt(prose); p != nil {
		t.Errorf("prose list read as a prompt: %+v", p.Options)
	}
	// At the bottom of the screen, where the input box was, it stands.
	if p := ParsePrompt("Pick one:\n1. Build\n2. Test\n"); p == nil || len(p.Options) != 2 {
		t.Errorf("bottom list: %+v", p)
	}
	if p := ParsePrompt("Pick one:\n1. Build\n2. Test\n\nNote.\nEnter to select · Esc to cancel\n"); p == nil || len(p.Options) != 2 {
		t.Errorf("keyed list: %+v", p)
	}
}

func derefStr(s *string) string {
	if s == nil {
		return "<nil>"
	}
	return *s
}

// Discord: BigXiaXia, 2026-12-10: agy's multiple choice ticks a box with
// Space; Enter answers the question. A pick sent Enter, so the question went
// by with nothing ticked.
func TestParsePromptAgyMultipleChoice(t *testing.T) {
	p := ParsePrompt(agyScreen(t, "multi-question.txt"))
	if p == nil || derefStr(p.Question) != "Question 1/2: Which fruits do you like?" || len(p.Options) != 4 || p.Cursor != 0 {
		t.Fatalf("multi-question: %+v", p)
	}
	if p.Options[0].Checked == nil || *p.Options[0].Checked || p.Options[3].Checked != nil {
		t.Errorf("boxes: %+v", p.Options)
	}
	if !p.SpaceToggles || p.ToggleKey() != "space" || !p.SubmitsByEnter() {
		t.Errorf("keys: space toggles %v, submits by Enter %v", p.SpaceToggles, p.SubmitsByEnter())
	}
	if derefStr(p.Hints) != "↑/↓ Navigate · → Next · space Toggle · enter Submit · esc Skip" {
		t.Errorf("hints %q", derefStr(p.Hints))
	}
	q := ParsePrompt(agyScreen(t, "question.txt"))
	if q == nil || q.SpaceToggles || q.ToggleKey() != "enter" || q.SubmitsByEnter() {
		t.Errorf("single choice: %+v", q)
	}
}

// X: @_Orion0o, 2026-12-10: a subagent's call waits on agy's approval panel
// over the input box. The box under it read as no question up, so the chat
// showed the turn finished, and a message sent met herdr-core's "is blocked
// (permission)".
func TestParsePromptAgySubagentApproval(t *testing.T) {
	s := agyScreen(t, "subagent-approval.txt")
	if InputBoxShows(s) {
		t.Error("input box taken for no question up")
	}
	if !ScreenDialog(s) {
		t.Error("approval panel not read as a dialog")
	}
	p := ParsePrompt(s)
	if p == nil || derefStr(p.Question) != "self needs approval for Bash" || len(p.Options) != 2 || p.Cursor != -1 {
		t.Fatalf("approval: %+v", p)
	}
	if p.Context == nil || p.Context.Title != "Bash" || derefStr(p.Context.Command) != "touch s5.txt" {
		t.Errorf("context: %+v", p.Context)
	}
	yes, no := p.OptionKeys("1"), p.OptionKeys("2")
	if len(yes) != 1 || yes[0][0] != "ctrl+k" || len(no) != 3 || no[0][0] != "alt+j" || no[1][0] != "2" || no[2][0] != "esc" {
		t.Errorf("keys: yes %v, no %v", yes, no)
	}
	// Without the subagents' list under the input box, too.
	bare := strings.Replace(s, "  ● Agent(self: S5 Shell Runner)  Blocked · Bash · 6s\n", "", 1)
	if InputBoxShows(bare) || ParsePrompt(bare) == nil {
		t.Error("panel over a bare input box not read")
	}
	// The panel's words in a reply, not over the input box, ask nothing.
	quoted := "┃ ctrl+k approve · alt+j manage\nthat is what it said.\n────────────────────\n> \n────────────────────\n? for shortcuts\n"
	if p := ParsePrompt(quoted); p != nil {
		t.Errorf("quoted panel read as a prompt: %+v", p)
	}
	if !InputBoxShows(quoted) {
		t.Error("quoted panel hid the input box")
	}
}

func TestParsePromptAgyFilePermission(t *testing.T) {
	s := agyScreen(t, "file-permission.txt")
	p := ParsePrompt(s)
	if p == nil || derefStr(p.Question) != "Allow creation of this file?" || len(p.Options) != 3 || p.Cursor != 0 || p.Options[2].Label != "No, deny creation" || p.Options[0].Keys != nil {
		t.Fatalf("file permission: %+v", p)
	}
	if InputBoxShows(s) {
		t.Error("input box seen in the dialog's place")
	}
}

func TestAgentBlocked(t *testing.T) {
	for _, err := range []error{
		&ChatAgentError{Msg: "t13 is blocked (permission)", Code: "agent_blocked"},
		&ChatAgentError{Msg: "The agent is waiting on a choice: answer the question on screen first.", Code: "agent_blocked"},
		&ChatAgentError{Msg: "t13 is blocked (permission)"},
		fmt.Errorf("send: %w", &ChatAgentError{Msg: "w1:t2 is blocked (auth)", Code: "blocked"}),
	} {
		if !AgentBlocked(err) {
			t.Errorf("%v: not read as blocked", err)
		}
	}
	for _, err := range []error{nil, errors.New("t13 is blocked (permission)"), &ChatAgentError{Msg: "The computer answered with HTTP 500."}} {
		if AgentBlocked(err) {
			t.Errorf("%v: read as blocked", err)
		}
	}
}

// X: @blankrezzz, 2026-12-13: agy 1.5.30's ask_question with long choices.
// agy wraps one back to the first column, or puts it all under its number
// when it doesn't fit beside it (Chinese). The choices read their first row
// only, or as a list without numbers with the keys line a sixth choice.
func TestParsePromptAgyWrappedChoices(t *testing.T) {
	for _, c := range []struct {
		name   string
		labels []string
	}{
		{"question-wrapped.txt", []string{
			"(Recommended) PostgreSQL - A powerful, open-source object-relational database system known for reliability, feature robustness, and ACID compliance.",
			"SQLite - A lightweight, serverless, self-contained SQL database engine ideal for local storage, embedded apps, and small-to-medium workloads.",
			"MySQL - A widely used open-source relational database management system optimized for high-read web applications and broad ecosystem support.",
			"DuckDB - An in-process analytical SQL database management system designed for fast OLAP queries on structured data.",
			"Write-in...",
		}},
		{"question-cjk.txt", []string{
			"(Recommended) 梳理当前工作区与代码结构：先快速浏览项目目录、关键配置文件与最近提交记录，明确当前上下文与待办事项。",
			"编写或运行自动化测试：针对核心模块补充单元测试或集成测试，并在合适的测试环境上运行验证，确保现有功能稳定可靠。",
			"排查并修复已知问题或性能瓶颈：定位近期出现的报错、边界情况或性能退化点，量化基线后再进行针对性的修复与优化。",
			"整理文档与发布准备：更新接口说明、使用指南或变更日志，检查配置与依赖项是否完整，为后续交付或合并做好准备。",
			"Write-in...",
		}},
	} {
		s := agyScreen(t, c.name)
		p := ParsePrompt(s)
		if p == nil || p.Bare || !strings.HasPrefix(derefStr(p.Question), "Question 1/1: ") || p.Cursor != 0 || !p.Cancel {
			t.Fatalf("%s: %+v", c.name, p)
		}
		var got []string
		for i, o := range p.Options {
			got = append(got, o.Label)
			if o.Number != fmt.Sprint(i+1) {
				t.Errorf("%s: option %d numbered %q", c.name, i, o.Number)
			}
		}
		if strings.Join(got, "\n") != strings.Join(c.labels, "\n") {
			t.Errorf("%s: labels\n%s\nwant\n%s", c.name, strings.Join(got, "\n"), strings.Join(c.labels, "\n"))
		}
		if derefStr(p.Hints) != "↑/↓ Navigate · enter Select · esc Skip" {
			t.Errorf("%s: hints %q", c.name, derefStr(p.Hints))
		}
		if !ScreenDialog(s) || InputBoxShows(s) {
			t.Errorf("%s: dialog %v, input box %v", c.name, ScreenDialog(s), InputBoxShows(s))
		}
	}
	// The call agy waits on has the choices word for word.
	p := ParsePrompt(agyScreen(t, "question-cjk.txt"))
	call := ToolCall{Name: "ask_user_question", Input: map[string]any{"questions": []any{map[string]any{
		"question": "下一步先做哪件事？",
		"options": []any{
			map[string]any{"label": "梳理当前工作区与代码结构"},
			map[string]any{"label": "编写或运行自动化测试：针对核心模块补充单元测试"},
			map[string]any{"label": "排查并修复已知问题或性能瓶颈：定位近期出现的报错"},
			"整理文档与发布准备：更新接口说明",
		},
		"multiSelect": false,
	}}}}
	a := AlignPrompt(p, []ToolCall{call})
	if derefStr(a.Question) != "下一步先做哪件事？" || a.Options[1].Label != "编写或运行自动化测试：针对核心模块补充单元测试" || a.Options[3].Label != "整理文档与发布准备：更新接口说明" || a.Options[4].Label != "Write-in..." || a.Cursor != 0 {
		t.Errorf("aligned: %q %+v", derefStr(a.Question), a.Options)
	}
}
