package turns

import (
	"reflect"
	"strings"
	"testing"
)

func TestUnsupportedParams(t *testing.T) {
	for _, c := range []struct {
		text string
		want []string
	}{
		// LiteLLM 1.115.1, a Responses request for an Anthropic, then a Chat one for a GPT it does not know yet.
		{`{"error":{"message":"litellm.UnsupportedParamsError: anthropic does not support parameters: ['prompt_cache_key'], for model=claude-sonnet-5-6. To drop these, set ` + "`litellm.drop_params=True`" + ` or for proxy:\n\n` + "`litellm_settings:\\n drop_params: true`" + `\n. Received Model Group=claude","type":"None","param":null,"code":"400"}}`, []string{"prompt_cache_key"}},
		{`openai does not support parameters: ['tool_choice', 'parallel_tool_calls'], for model=gpt-6.3`, []string{"tool_choice", "parallel_tool_calls"}},
		{`ollama does not support parameters: {'tool_choice': 'auto'}, for model=q`, []string{"tool_choice"}},
		{`{"error":{"message":"Unsupported parameter: 'reasoning_effort' is not supported with this model.","param":"reasoning_effort","code":"unsupported_parameter"}}`, []string{"reasoning_effort"}},
		{`Unsupported parameter: 'reasoning.summary' is not supported with this model.`, []string{"reasoning.summary"}},
		{`Unrecognized request argument supplied: prompt_cache_key`, []string{"prompt_cache_key"}},
		{`Unsupported parameter(s): ` + "`store`", []string{"store"}},
		{`Invalid JSON payload received. Unknown name \"prompt_cache_key\": Cannot find field.`, []string{"prompt_cache_key"}},
		{`json: unknown field \"store\"`, []string{"store"}},
		{`property 'store' is unsupported`, []string{"store"}},
		{`{"detail":[{"type":"extra_forbidden","loc":["body","store"],"msg":"Extra inputs are not permitted","input":false}]}`, []string{"store"}},
		{`prompt_cache_key: Extra inputs are not permitted`, []string{"prompt_cache_key"}},
		// A refused value, a field a reply needs, a field that is not Alma's to drop.
		{`Unsupported value: 'reasoning_effort' does not support 'xhigh' with this model. Supported values are: 'low', 'medium', and 'high'.`, nil},
		{`anthropic does not support parameters: ['tools', 'temperature'], for model=x`, nil},
		{`messages[0].content: Extra inputs are not permitted; store was fine`, nil},
		{`This model's maximum context length is 8192 tokens.`, nil},
	} {
		got := unsupportedParams(c.text)
		seen := map[string]bool{}
		var uniq []string
		for _, n := range got {
			if !seen[n] {
				seen[n], uniq = true, append(uniq, n)
			}
		}
		if !reflect.DeepEqual(uniq, c.want) {
			t.Errorf("%.90s: %v, want %v", c.text, uniq, c.want)
		}
	}
}

func TestRefusedParams(t *testing.T) {
	resetRefusedParams()
	t.Cleanup(resetRefusedParams)
	const url = "http://gw.test/v1/responses"
	names := []string{"prompt_cache_key", "store"}
	up := &ccUpstream{refuse: func(b string) (int, string) {
		for _, n := range names { // one field a request
			if strings.Contains(b, `"`+n+`"`) {
				return 400, `{"error":{"message":"litellm.UnsupportedParamsError: x does not support parameters: ['` + n + `'], for model=m"}}`
			}
		}
		return 0, ""
	}}
	body := `{"model":"m","input":[{"role":"user","content":"say \"store\" & <b>"}],"store":false,"prompt_cache_key":"t1","tool_choice":"auto"}`
	f := RefusedParams("m", up.fetch)
	if st, _ := ccPost(t, f, url, body); st != 200 {
		t.Fatalf("status %d", st)
	}
	if got := up.got(); len(got) != 3 || got[0] != body || got[2] != `{"model":"m","input":[{"role":"user","content":"say \"store\" & <b>"}],"tool_choice":"auto"}` {
		t.Fatalf("sent %q", got)
	}
	// Known from now on, for that model there and no other.
	if ccPost(t, f, url, body); len(up.got()) != 4 {
		t.Fatalf("asked again: %q", up.got())
	}
	names = nil
	if ccPost(t, RefusedParams("n", up.fetch), url, body); up.got()[4] != body {
		t.Fatalf("another model lost its fields: %s", up.got()[4])
	}
}

func TestRefusedParamsLeavesOtherErrors(t *testing.T) {
	resetRefusedParams()
	t.Cleanup(resetRefusedParams)
	const url = "http://gw.test/v1/chat/completions"
	for _, c := range []struct {
		status     int
		body, text string
	}{
		{400, `{"model":"m","tool_choice":{"type":"function"}}`, `does not support parameters: ['tool_choice']`}, // a tool was asked for
		{400, `{"model":"m"}`, `does not support parameters: ['store']`},                                         // not ours: from an Extra Body
		{429, `{"model":"m","store":true}`, `does not support parameters: ['store']`},
		{400, `{"model":"m","store":true}`, `context length exceeded`},
	} {
		up := &ccUpstream{refuse: func(string) (int, string) { return c.status, c.text }}
		st, text := ccPost(t, RefusedParams("m", up.fetch), url, c.body)
		if st != c.status || text != c.text || len(up.got()) != 1 {
			t.Errorf("%s: %d %q after %d requests", c.body, st, text, len(up.got()))
		}
	}
	// An API that refuses for ever is not asked for ever.
	up := &ccUpstream{refuse: func(string) (int, string) { return 400, `Unknown parameter: 'reasoning'` }}
	if st, _ := ccPost(t, RefusedParams("m", up.fetch), url, `{"model":"m","reasoning":{"effort":"low"}}`); st != 400 || len(up.got()) != 2 {
		t.Errorf("%d after %d requests", st, len(up.got()))
	}
}
