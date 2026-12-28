package turnprep

import (
	"os"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// The cases electron/plainChat.test.ts reads too.
func TestPlainChat(t *testing.T) {
	raw, err := os.ReadFile("testdata/plainchat.json")
	if err != nil {
		t.Fatal(err)
	}
	v, err := jsonx.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	cases, _ := v.([]any)
	if len(cases) < 15 {
		t.Fatalf("%d cases", len(cases))
	}
	for _, c := range cases {
		co, _ := jsonx.AsObject(c)
		req, _ := jsonx.AsObject(co.Val("req"))
		on := func(k string) bool { return req.Val(k) == true }
		in := PlainChatInputs{ToolKeys: req.Val("toolKeys"), EnabledMCP: req.Val("enabledMCPServerIds"), HasSource: req.Has("source"),
			ACP: on("acp"), Headless: on("headless"), Isolated: on("isolated"), Cron: on("cron"), Lead: on("lead"),
			Artifacts: on("artifacts"), ThreadSkillIDs: req.Val("threadSkillIds"), Claude: on("claude")}
		list, _ := req.Val("messages").([]any)
		for _, m := range list {
			mo, _ := jsonx.AsObject(m)
			in.Messages = append(in.Messages, mo)
		}
		if got := PlainChat(in); got != (co.Val("plain") == true) {
			t.Errorf("%s: plain = %v", co.Val("name"), got)
		}
	}
}

func TestClaudeModel(t *testing.T) {
	for _, c := range []struct {
		typ, format, model string
		want               bool
	}{
		{"anthropic", "", "any", true},
		{"claude-subscription", "", "any", true},
		{"custom", "anthropic", "any", true},
		{"custom", "openai-chat", "qwen4", false},
		{"openrouter", "", "anthropic/Claude-Sonnet-5", true},
		{"ollama", "", "qwen4", false},
	} {
		if got := ClaudeModel(c.typ, c.format, c.model); got != c.want {
			t.Errorf("%+v: %v", c, got)
		}
	}
}
