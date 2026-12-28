package turnprep

import (
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func TestSkillsBody(t *testing.T) {
	base := func() SkillsBodyInputs {
		return SkillsBodyInputs{ThreadID: "t1", WorkspacePath: "/w", HasThread: true, RawUserText: "make slides",
			Enabled: []OfferedSkill{{ID: "a", Name: "A", Offered: true}, {ID: "h", Name: "herdr", Offered: false}}}
	}
	ans := func(s string) *SkillsAnalysis {
		v, err := jsonx.Parse([]byte(s))
		if err != nil {
			t.Fatal(err)
		}
		return &SkillsAnalysis{Asked: true, Answer: v}
	}

	in := base()
	in.Analysis = ans(`{"result":{"skillIds":["a"]}}`)
	b := SkillsBody(in)
	want := `{"threadId":"t1","workspacePath":"/w","hasThread":true,"auto":true,"analysisSkillIds":["a"],"presentation":true,"threadSkillIds":null,"defaultSkillSelection":"auto","hideOtherSkills":false,"allow":null,"forceNoTools":false,"acp":false,"enabledIds":["a"],"unofferedIds":["h"]}`
	if b.Why != "" || string(jsonx.Marshal(b.Value)) != want {
		t.Fatalf("got %s (%s)\nwant %s", jsonx.Marshal(b.Value), b.Why, want)
	}

	// A timeout and a null result give no ids; a fallback is Node's.
	for s, why := range map[string]string{`{"timeout":true}`: "", `{"result":null}`: "", `{"fallback":"off"}`: "fallback"} {
		in := base()
		in.Analysis = ans(s)
		b := SkillsBody(in)
		if why != "" {
			if !strings.Contains(b.Why, why) {
				t.Errorf("%s: want not built, got %q", s, b.Why)
			}
			continue
		}
		if b.Why != "" || obj(b.Value).Val("analysisSkillIds") != nil {
			t.Errorf("%s: got %s (%s)", s, jsonx.Marshal(b.Value), b.Why)
		}
	}
	// Auto with offered skills and no Go analysis: Node ran it.
	if b := SkillsBody(base()); b.Why == "" {
		t.Error("an analysis Node ran: want not built")
	}
	// With no tool model Node's analysis answers no skills.
	in = base()
	in.NoToolModel = true
	if b := SkillsBody(in); b.Why != "" || string(jsonx.Marshal(obj(b.Value).Val("analysisSkillIds"))) != "[]" {
		t.Errorf("no tool model: %s (%s)", jsonx.Marshal(b.Value), b.Why)
	}
	// The thread's own picks: not auto, no analysis, no presentation.
	in = base()
	in.ThreadSkillIDs = []any{"a"}
	b = SkillsBody(in)
	if b.Why != "" || obj(b.Value).Val("auto") != false || obj(b.Value).Val("presentation") != false {
		t.Fatalf("explicit picks: %s (%s)", jsonx.Marshal(b.Value), b.Why)
	}
	// A cron thread is never auto; a non-string default reads ''.
	in = base()
	in.Cron = true
	in.DefaultSelection = 3.0
	b = SkillsBody(in)
	if b.Why != "" || obj(b.Value).Val("auto") != false || obj(b.Value).Val("defaultSkillSelection") != "" {
		t.Fatalf("cron: %s (%s)", jsonx.Marshal(b.Value), b.Why)
	}
	// An allow-list with none of the offered skills: no analysis to run.
	in = base()
	in.Allow = []string{"zzz"}
	b = SkillsBody(in)
	if b.Why != "" || string(jsonx.Marshal(obj(b.Value).Val("allow"))) != `["zzz"]` {
		t.Fatalf("allow: %s (%s)", jsonx.Marshal(b.Value), b.Why)
	}
	// No typed text under auto: Node may not have reloaded.
	in = base()
	in.RawUserText = "  "
	if b := SkillsBody(in); b.Why == "" {
		t.Error("empty text: want not built")
	}
	if l, ok := AllowList([]string{"Pdf", "pdf", "Docx"}); !ok || strings.Join(l, ",") != "pdf,docx" {
		t.Errorf("AllowList: %v %v", l, ok)
	}
	if _, ok := AllowList([]string{"Éa"}); ok {
		t.Error("AllowList: non-ASCII wants Node")
	}
}

func obj(v any) *jsonx.Object { o, _ := jsonx.AsObject(v); return o }

func TestAutoSkills(t *testing.T) {
	for _, c := range []struct {
		ids, def any
		want     bool
	}{
		{AutoSkillSelection, "auto", true}, {AutoSkillSelection, "none", true}, {AutoSkillSelection, "all", true},
		{nil, nil, true}, {nil, "auto", true}, {nil, "none", false}, {nil, "all", false},
		// Chats of a desktop that wrote the tools' marker.
		{"__auto__", nil, true}, {"__auto__", "auto", true}, {"__auto__", "none", true}, {"__auto__", "all", false},
		{[]any{}, "auto", false}, {[]any{"a"}, "auto", false},
	} {
		if got := AutoSkills(c.ids, c.def); got != c.want {
			t.Errorf("AutoSkills(%v, %v) = %v", c.ids, c.def, got)
		}
	}
}
