package turnprep

import (
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func parse(t *testing.T, s string) *jsonx.Object {
	t.Helper()
	v, err := jsonx.Parse([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	o, _ := jsonx.AsObject(v)
	return o
}

const base = `"prompt":{"result":{"systemPrompt":"BASE","dynamicContext":"DYN","fileMemoryContext":"F"}}`

func TestComposeHead(t *testing.T) {
	guide := parse(t, `{"result":{"prompt":"+GUIDE","clues":"\n\nCLUES"}}`)
	for _, tc := range []struct {
		name, prompt, sys, dyn, once, why string
	}{
		{"all", `{` + base + `,"skills":{"result":{"skillIds":["a"],"prompt":"+SK"}},"channel":{"result":{"system":"+CH","dynamic":"+CD"}},"project":{"result":"PROJ"},"refs":{"result":"REFS"}}`,
			"BASE+GUIDE+SK+CH\n\nPROJ", "DYN+CD", "<time_clues>\nCLUES\n</time_clues>|REFS", ""},
		{"picks, time clues and references are once blocks", `{` + base + `,"skills":{"result":{"skillIds":["a"],"prompt":"+SK","picked":"<available_skills>\nA\n</available_skills>"}},"project":{"result":""},"refs":{"result":"<referenced_objects>\nRULES\n\nCARDS\n\nMORE\n</referenced_objects>"}}`,
			"BASE+GUIDE+SK", "DYN", "<available_skills>\nA\n</available_skills>|<time_clues>\nCLUES\n</time_clues>|<reference_rules>\nRULES\n</reference_rules>|<referenced_objects>\nCARDS\n\nMORE\n</referenced_objects>", ""},
		{"the prompt's own once blocks come first", `{"prompt":{"result":{"systemPrompt":"BASE","dynamicContext":"DYN","fileMemoryContext":"F","once":["<emotion_rules>\nE\n</emotion_rules>","<fatigue_rules>\nT\n</fatigue_rules>"]}},"skills":{"result":{"skillIds":["a"],"prompt":"+SK","picked":"<available_skills>\nA\n</available_skills>"}},"project":{"result":""},"refs":{"result":""}}`,
			"BASE+GUIDE+SK", "DYN", "<emotion_rules>\nE\n</emotion_rules>|<fatigue_rules>\nT\n</fatigue_rules>|<available_skills>\nA\n</available_skills>|<time_clues>\nCLUES\n</time_clues>", ""},
		{"no skills picked, empty card and refs, no channel", `{` + base + `,"skills":{"result":{"skillIds":[],"prompt":""}},"project":{"result":""},"refs":{"result":""}}`,
			"BASE+GUIDE", "DYN", "<time_clues>\nCLUES\n</time_clues>", ""},
		{"auto mode with no always-inject skills still appends other_skills", `{` + base + `,"skills":{"result":{"skillIds":[],"prompt":"\n\n<other_skills>\nX\n</other_skills>"}},"project":{"result":""},"refs":{"result":""}}`,
			"BASE+GUIDE\n\n<other_skills>\nX\n</other_skills>", "DYN", "<time_clues>\nCLUES\n</time_clues>", ""},
		{"skills fell back", `{` + base + `,"skills":{"fallback":"x"},"project":{"result":""},"refs":{"result":""}}`, "", "", "", "skills"},
		{"refs not asked", `{` + base + `,"skills":{"result":{"skillIds":[],"prompt":""}},"project":{"result":""}}`, "", "", "", "refs"},
		{"channel fell back", `{` + base + `,"skills":{"result":{"skillIds":[],"prompt":""}},"channel":{"fallback":"x"},"project":{"result":""},"refs":{"result":""}}`, "", "", "", "channel"},
		{"no base", `{"skills":{"result":{"skillIds":[],"prompt":""}}}`, "", "", "", "prompt"},
	} {
		h, why := ComposeHead(parse(t, tc.prompt), guide)
		if why != tc.why {
			t.Errorf("%s: why %q, want %q", tc.name, why, tc.why)
			continue
		}
		if why != "" {
			if h != nil {
				t.Errorf("%s: head with a fallback", tc.name)
			}
			continue
		}
		if h.SystemPrompt != tc.sys || h.DynamicContext != tc.dyn || strings.Join(h.Once, "|") != tc.once {
			t.Errorf("%s: got %q / %q / %q", tc.name, h.SystemPrompt, h.DynamicContext, h.Once)
		}
	}
	if _, why := ComposeHead(parse(t, `{`+base+`}`), parse(t, `{"fallback":"x","toolSearch":true}`)); why != "guide" {
		t.Errorf("guide fallback: why %q", why)
	}
	if _, why := ComposeHead(parse(t, `{`+base+`}`), nil); why != "guide" {
		t.Errorf("no guide: why %q", why)
	}
}

// The bytes Node's compareGoHead reads.
func TestHeadAnswerBytes(t *testing.T) {
	h := &Head{SystemPrompt: "a\n\"b\"", DynamicContext: "", Once: []string{"<a>"}}
	if got := string(jsonx.Marshal(h.Answer(""))); got != `{"result":{"systemPrompt":"a\n\"b\"","dynamicContext":"","once":["<a>"]}}` {
		t.Errorf("result: %s", got)
	}
	if got := string(jsonx.Marshal((*Head)(nil).Answer("skills"))); got != `{"fallback":"skills"}` {
		t.Errorf("fallback: %s", got)
	}
}

func TestHeadsTakeOnce(t *testing.T) {
	var h Heads
	if p := h.Take("x"); p != nil {
		t.Fatal("empty store")
	}
	o := jsonx.NewObject()
	h.Put("x", o)
	if p := h.Take("x"); p != o {
		t.Fatal("take")
	}
	if p := h.Take("x"); p != nil {
		t.Fatal("take once")
	}
}

func TestEnabledKillSwitches(t *testing.T) {
	for _, k := range []string{"ALMA_NODE_GEN_PREPARE", "ALMA_NODE_GEN_OWNER", "ALMA_NODE_GEN_REGISTRY"} {
		t.Setenv(k, "1")
		if Enabled() {
			t.Errorf("%s=1: enabled", k)
		}
		t.Setenv(k, "")
	}
	if !Enabled() {
		t.Error("not enabled")
	}
}
