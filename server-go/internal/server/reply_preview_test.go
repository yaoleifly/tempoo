package server

import (
	"context"
	"strings"
	"testing"
)

func TestReplyNotifyFinalPhaseAndThinkTags(t *testing.T) {
	s, db, sent := pushServer(t)
	ctx := context.Background()
	t.Setenv("ALMA_MOBILE_PUSH_IGNORE_IDLE", "1")
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO chat_threads (id, title) VALUES ('t1', 'Build')`)
	exec(`INSERT INTO chat_messages (id, message) VALUES
		('single', ?),
		('multistep', ?),
		('tool_only_with_pretext', ?),
		('dynamic_tool_only', ?),
		('completion_out', ?),
		('completion_in', ?),
		('completion_empty', ?),
		('sentinel_then_tool', ?),
		('tool_only', ?),
		('conclusion_then_code', ?),
		('inline_think', ?),
		('unclosed_think_then_text', ?),
		('prose_and_fence_think', ?),
		('xmas_and_pair', ?)`,
		`{"role":"assistant","parts":[{"type":"step-start"},{"type":"reasoning","text":"hmm"},{"type":"text","text":"All checks passed."}]}`,
		`{"role":"assistant","parts":[{"type":"step-start"},{"type":"text","text":"Let me check the logs first."},{"type":"tool-Bash","input":{}},{"type":"step-start"},{"type":"text","text":"Patching the handler now."},{"type":"dynamic-tool","toolName":"Edit","input":{}},{"type":"step-start"},{"type":"reasoning","text":"verify"},{"type":"text","text":"Fixed the login crash.\n\nChanged:\n- auth.go"}]}`,
		`{"role":"assistant","parts":[{"type":"step-start"},{"type":"text","text":"Running the migration script..."},{"type":"tool-Bash","input":{}}]}`,
		`{"role":"assistant","parts":[{"type":"text","text":"Checking status..."},{"type":"dynamic-tool","toolName":"mcp_status","input":{}}]}`,
		`{"role":"assistant","parts":[{"type":"text","text":"Inspecting files..."},{"type":"tool-Read","input":{}},{"type":"tool-AttemptCompletion","input":{"result":"fallback"},"output":{"result":"Done: updated 2 configs.\n\nDetails follow."}}]}`,
		`{"role":"assistant","parts":[{"type":"text","text":"Working..."},{"type":"tool-AttemptCompletion","input":{"result":"All set."}}]}`,
		`{"role":"assistant","parts":[{"type":"text","text":"Working..."},{"type":"tool-AttemptCompletion","input":{},"output":{}}]}`,
		`{"role":"assistant","parts":[{"type":"text","text":"(no output)"},{"type":"tool-Bash","input":{}}]}`,
		`{"role":"assistant","parts":[{"type":"step-start"},{"type":"tool-Bash","input":{}}]}`,
		`{"role":"assistant","parts":[{"type":"text","text":"Fixed in 3 files.\n\n`+"```go\\nreturn nil\\n```"+`\n\n- a.go"}]}`,
		`{"role":"assistant","parts":[{"type":"text","text":"Checking..."},{"type":"tool-Read","input":{}},{"type":"text","text":"<thought>Summarize concisely.</thought>\n\nDeployed v1.2.\n\nDetails"}]}`,
		`{"role":"assistant","parts":[{"type":"text","text":"<think>unclosed draft"},{"type":"text","text":"Actual conclusion."}]}`,
		`{"role":"assistant","parts":[{"type":"text","text":"Use `+"`<think>`"+` tags or <thought> blocks carefully."}]}`,
		`{"role":"assistant","parts":[{"type":"text","text":"<span christmas></span>\n\n`+strings.Repeat("a", 109)+`🎉tail"}]}`,
	)

	cases := []struct {
		msg      string
		overview string
	}{
		{"single", ""},
		{"multistep", ""},
		{"tool_only_with_pretext", ""},
		{"dynamic_tool_only", ""},
		{"completion_out", ""},
		{"completion_in", ""},
		{"completion_empty", ""},
		{"sentinel_then_tool", ""},
		{"tool_only", ""},
		{"conclusion_then_code", ""},
		{"inline_think", ""},
		{"unclosed_think_then_text", ""},
		{"prose_and_fence_think", ""},
		{"xmas_and_pair", ""},
		{"multistep", "  Custom overview wins  "},
	}
	for _, c := range cases {
		if err := s.replyNotifyGo(ctx, db, "t1", c.msg, c.overview); err != nil {
			t.Fatalf("%s: %v", c.msg, err)
		}
	}

	want := []string{
		"reply|Build|All checks passed.",
		"reply|Build|Fixed the login crash.",
		"reply|Build|Running the migration script...",
		"reply|Build|Checking status...",
		"reply|Build|Done: updated 2 configs.",
		"reply|Build|All set.",
		"reply|Build|Working...",
		"reply|Build|Fixed in 3 files.",
		"reply|Build|Deployed v1.2.",
		"reply|Build|Actual conclusion.",
		"reply|Build|Use `<think>` tags or <thought> blocks carefully.",
		"reply|Build|" + strings.Repeat("a", 109) + "…",
		"reply|Build|Custom overview wins",
	}
	if got := strings.Join(*sent, "\n"); got != strings.Join(want, "\n") {
		t.Fatalf("sent\n%s\n\nwant\n%s", got, strings.Join(want, "\n"))
	}
}

func TestStripInlineThinkTags(t *testing.T) {
	for _, c := range []struct {
		name string
		in   string
		want string
	}{
		{"think block", "<think>plan</think>\n\nFinal answer.", "Final answer."},
		{"thinking multiline", "<thinking>step 1\nstep 2</thinking>\nFixed 3 bugs.", "Fixed 3 bugs."},
		{"thought inline follow", "<thought>checking</thought>Done.", "Done."},
		{"uppercase and crlf", "  <THINK>upper</THINK>\r\nResult: OK", "Result: OK"},
		{"unicode case length safety", "<think>İstanbul plan</think>\nİstanbul ready.", "İstanbul ready."},
		{"chained blocks", "<think>a</think> <thought>b</thought>Answer.", "Answer."},
		{"unclosed to eof", "<think>still thinking...", ""},
		{"inline mention preserved", "Use `<think>` tags or <thought> blocks.", "Use `<think>` tags or <thought> blocks."},
		{"backtick fence preserved", "```xml\n<think>example</think>\n```\n\nSummary.", "```xml\n<think>example</think>\n```\n\nSummary."},
		{"tilde fence preserved", "~~~\n<thought>sample</thought>\n~~~", "~~~\n<thought>sample</thought>\n~~~"},
	} {
		if got := stripInlineThinkTags(c.in); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestPreviewClampSurrogatePair(t *testing.T) {
	exact := strings.Repeat("a", 110)
	if got := previewClamp(exact); got != exact {
		t.Fatalf("exact 110: got %q", got)
	}
	// 109 BMP + astral emoji (2 UTF-16 units) -> splits at 110, drops lone high surrogate.
	split := strings.Repeat("a", 109) + "🎉tail"
	if got, want := previewClamp(split), strings.Repeat("a", 109)+"…"; got != want {
		t.Fatalf("split pair: got %q, want %q", got, want)
	}
	// 108 BMP + astral emoji (ends right at 110) + tail -> keeps emoji intact.
	fits := strings.Repeat("a", 108) + "🎉tail"
	if got, want := previewClamp(fits), strings.Repeat("a", 108)+"🎉…"; got != want {
		t.Fatalf("pair fits: got %q, want %q", got, want)
	}
}
