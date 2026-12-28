package turns

import (
	"net/http"
	"strings"
	"testing"
)

// The same table as electron/thinking-off.test.ts.
func TestThinkingOffFields(t *testing.T) {
	const disabled, qwen = `{"thinking":{"type":"disabled"}}`, `{"enable_thinking":false}`
	for _, c := range []struct{ model, want string }{
		{"deepseek-v4.1-flash", disabled},
		{"workbuddy-ai/deepseek-v4.1-flash", disabled},
		{"DeepSeek-V3.2", disabled},
		{"deepseek-reasoner", ""},
		{"deepseek-r1", ""},
		{"deepseek-r1-distill-qwen3-8b", ""},
		{"glm-4.5-air", disabled},
		{"glm-5", disabled},
		{"z-ai/glm-5.2", disabled},
		{"glm-5-2-260617", disabled},
		{"glm-5p1", disabled},
		{"glm-5.3-flash", ""},
		{"glm-5-4-260901", ""},
		{"glm-6", ""},
		{"glm-4-9b-chat", ""},
		{"glm-4-0520", ""},
		{"chatglm3-6b", ""},
		{"doubao-seed-2-1-pro-260715", disabled},
		{"doubao-seed-1-6-thinking-250715", ""},
		{"doubao-1-5-pro-32k", ""},
		{"qwen3.8-plus", qwen},
		{"Qwen/Qwen3-32B", qwen},
		{"qwen-plus-latest", qwen},
		{"qwen3-next-80b-a3b-thinking", ""},
		{"qwq-32b", ""},
		{"qwen2.5-72b-instruct", ""},
		{"kimi-k3", ""},
		{"minimax-m3", ""},
		{"gpt-5.2", ""},
		{"claude-opus-5-6", ""},
		{"", ""},
	} {
		got := ""
		if o := thinkingOffFields(c.model); o != nil {
			b, _ := o.MarshalJSON()
			got = string(b)
		}
		if got != c.want {
			t.Errorf("%s: %s, want %s", c.model, got, c.want)
		}
	}
}

// A model that cannot stop thinking: the off switch goes, and only that.
func TestRefusedOffSwitch(t *testing.T) {
	t.Cleanup(resetRefusedParams)
	const url = "http://gw.test/v1/chat/completions"
	for _, c := range []struct{ off, on, text string }{
		{`"thinking":{"type":"disabled"}`, `"reasoning_effort":"high"`, `This model only supports thinking mode.`},
		{`"enable_thinking":false`, `"enable_thinking":true`, `parameter.enable_thinking must be set to true`},
		{`"reasoning":{"effort":"none"}`, `"reasoning":{"effort":"high"}`, `Unsupported value: 'none' is not supported`},
	} {
		resetRefusedParams()
		up := &ccUpstream{refuse: func(b string) (int, string) {
			if strings.Contains(b, c.off) {
				return http.StatusBadRequest, c.text
			}
			return 0, ""
		}}
		f := RefusedParams("deepseek-v9", up.fetch)
		if st, _ := ccPost(t, f, url, `{"model":"m",`+c.off+`}`); st != 200 || up.got()[1] != `{"model":"m"}` {
			t.Fatalf("%s: %d %q", c.off, st, up.got())
		}
		ccPost(t, f, url, `{"model":"m",`+c.off+`}`)
		ccPost(t, f, url, `{"model":"m",`+c.on+`}`)
		if got := up.got(); len(got) != 4 || got[3] != `{"model":"m",`+c.on+`}` {
			t.Errorf("%s: sent %q", c.off, got)
		}
	}
	// An error about something else is the user's to see.
	resetRefusedParams()
	up := &ccUpstream{refuse: func(string) (int, string) { return 400, `context length exceeded` }}
	if st, _ := ccPost(t, RefusedParams("deepseek-v4", up.fetch), url, `{"thinking":{"type":"disabled"}}`); st != 400 || len(up.got()) != 1 {
		t.Errorf("%d after %d requests", st, len(up.got()))
	}
}
