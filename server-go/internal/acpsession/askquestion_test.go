package acpsession

import (
	"reflect"
	"testing"

	"github.com/yetone/alma/server-go/ai/jsjson"
)

func decode(t *testing.T, s string) any {
	t.Helper()
	v, err := jsjson.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestParseElicitationTwoQuestions(t *testing.T) {
	req := decode(t, `{"mode":"form","message":"Answer these","requestedSchema":{"type":"object","properties":{
		"question_1":{"type":"string","title":"Lang","description":"Which language?","oneOf":[
			{"const":"Go","title":"Go — fast builds"},
			{"const":"Rust","title":"Rust","_meta":{"_claude/askUserQuestionOption":{"description":"safe","preview":"fn main(){}"}}}]},
		"question_1_custom":{"type":"string","title":"Other"},
		"question_0":{"type":"array","title":"Tools","description":"Which tools?","items":{"anyOf":[{"const":"vim"},{"const":"emacs","title":"emacs — an OS"}]}}}}}`)
	p := ParseElicitation(req)
	if p == nil {
		t.Fatal("nil")
	}
	if !reflect.DeepEqual(p.FieldKeys, []string{"question_1", "question_0"}) || *p.CustomFieldKeys[0] != "question_1_custom" || p.CustomFieldKeys[1] != nil {
		t.Fatalf("%v %v", p.FieldKeys, p.CustomFieldKeys)
	}
	q0, q1 := p.Questions[0], p.Questions[1]
	if q0.Question != "Which language?" || q0.Header != "Lang" || q0.MultiSelect || !q0.AllowCustomAnswer {
		t.Fatalf("%+v", q0)
	}
	if !reflect.DeepEqual(q0.Options, []QuestionOption{{Label: "Go", Description: "fast builds"}, {Label: "Rust", Description: "safe", Preview: "fn main(){}"}}) {
		t.Fatalf("%+v", q0.Options)
	}
	if !q1.MultiSelect || !q1.AllowCustomAnswer || q1.Options[1].Description != "an OS" {
		t.Fatalf("%+v", q1)
	}
	content := ElicitationResponseContent(p, []QuestionAnswer{{Selected: []string{"Go"}, Custom: "  Zig "}, {Selected: []string{"vim", "", "emacs"}}})
	if got := jsjson.MarshalString(content); got != `{"question_1_custom":"Zig","question_0":["vim","emacs"]}` {
		t.Fatal(got)
	}
	content = ElicitationResponseContent(p, []QuestionAnswer{{Selected: []string{"Rust", "Go"}}})
	if got := jsjson.MarshalString(content); got != `{"question_1":"Rust"}` {
		t.Fatal(got)
	}
}

func TestParseElicitationSingleAndRejects(t *testing.T) {
	p := ParseElicitation(decode(t, `{"mode":"form","message":"Pick one","requestedSchema":{"properties":{"q":{"title":"H","description":"D","enum":["a","b"]}}}}`))
	if p == nil || p.Questions[0].Question != "Pick one" || p.Questions[0].AllowCustomAnswer || len(p.Questions[0].Options) != 2 {
		t.Fatalf("%+v", p)
	}
	for _, s := range []string{
		`{"mode":"url","url":"https://x"}`,
		`{"mode":"form","requestedSchema":{"properties":{"name":{"type":"string"}}}}`,
		`{"mode":"form"}`,
		`"x"`,
	} {
		if ParseElicitation(decode(t, s)) != nil {
			t.Fatal(s)
		}
	}
}

// agy-acp 0.5.2's ask_question: a form a question, the question as title and
// message (X: @Karmiator).
func TestParseElicitationAgyAcp(t *testing.T) {
	form := func(message, key, prop string) *ParsedQuestion {
		t.Helper()
		p := ParseElicitation(decode(t, `{"mode":"form","message":"`+message+`","requestedSchema":{"type":"object","properties":{"`+key+`":`+prop+`},"required":["`+key+`"]}}`))
		if p == nil || len(p.Questions) != 1 {
			t.Fatalf("%s: %+v", message, p)
		}
		return p
	}
	p := form("Ship it?", "q0", `{"type":"string","title":"Ship it?","oneOf":[{"const":"Yes","title":"Yes"},{"const":"No","title":"No"}]}`)
	if q := p.Questions[0]; q.Header != "" || q.Question != "Ship it?" || q.AllowCustomAnswer || len(q.Options) != 2 {
		t.Fatalf("%+v", q)
	}
	p = form("[Question 2/2] Which parts?", "q1", `{"type":"array","title":"Which parts?","items":{"anyOf":[{"const":"a","title":"a"},{"const":"b","title":"b"}]}}`)
	if q := p.Questions[0]; q.Header != "" || q.Question != "[Question 2/2] Which parts?" || !q.MultiSelect {
		t.Fatalf("%+v", q)
	}
	// Without options there is only an answer to type.
	p = form("What name?", "q0", `{"type":"string","title":"What name?"}`)
	if q := p.Questions[0]; q.Header != "" || q.Question != "What name?" || !q.AllowCustomAnswer || q.Options == nil || len(q.Options) != 0 {
		t.Fatalf("%+v", q)
	}
	if got := jsjson.MarshalString(ElicitationResponseContent(p, []QuestionAnswer{{Custom: "alma"}})); got != `{"q0":"alma"}` {
		t.Fatal(got)
	}
	if ParseElicitation(decode(t, `{"mode":"form","message":"Sign in","requestedSchema":{"properties":{"password":{"type":"string","title":"Password"}}}}`)) != nil {
		t.Fatal("a form of plain fields")
	}
}

func TestParsePermissionMetaClaude(t *testing.T) {
	p := ParsePermissionMeta(decode(t, `{"claudeCode":{"askUserQuestion":{"allowCustomAnswer":true,"questions":[
		{"question":"Q1?","header":"Same","multiSelect":true,"options":[{"label":"a","description":"A"}]},
		{"question":"Q1?","header":"Same","options":[{"label":"b"}]},
		{"question":"Q3?","header":"H3","options":[]}]}}}`))
	if p == nil || p.Source != "claude" || p.Kind != "permission" {
		t.Fatalf("%+v", p)
	}
	if !reflect.DeepEqual(p.AnswerKeys, []string{"0", "1", "Q3?"}) || !p.Questions[0].MultiSelect || !p.Questions[1].AllowCustomAnswer {
		t.Fatalf("%+v", p)
	}
	meta := PermissionOutcomeMeta(p, []QuestionAnswer{{Selected: []string{"a"}}, {}, {Custom: "mine"}})
	if got := jsjson.MarshalString(meta); got != `{"claudeCode":{"askUserQuestion":{"answers":{"0":["a"],"Q3?":"mine"}}}}` {
		t.Fatal(got)
	}
	if ParsePermissionMeta(decode(t, `{"claudeCode":{"askUserQuestion":{"questions":[{"question":"q","header":"h","options":[{"label":5}]}]}}}`)) != nil {
		t.Fatal("bad option accepted")
	}
}

func TestParsePermissionMetaCodex(t *testing.T) {
	p := ParsePermissionMeta(decode(t, `{"codex":{"requestUserInput":{"questions":[
		{"id":"tok","question":"Token?","header":"Auth","is_secret":true,"isOther":true},
		{"id":"env","question":"Env?","header":"Env","options":[{"label":"prod"},{"label":"dev"}]}]}}}`))
	if p == nil || p.Source != "codex" || !*p.Questions[0].IsSecret || !p.Questions[0].AllowCustomAnswer || p.Questions[1].MultiSelect {
		t.Fatalf("%+v", p)
	}
	if !reflect.DeepEqual(p.AnswerKeys, []string{"tok", "env"}) {
		t.Fatal(p.AnswerKeys)
	}
	meta := PermissionOutcomeMeta(p, []QuestionAnswer{{Custom: "s3cret"}, {Selected: []string{"dev"}}})
	if got := jsjson.MarshalString(meta); got != `{"codex":{"requestUserInput":{"answers":{"tok":{"answers":["s3cret"]},"env":{"answers":["dev"]}}}}}` {
		t.Fatal(got)
	}
	if ParsePermissionMeta(decode(t, `{"codex":{"requestUserInput":{"questions":[{"id":"x","question":"q","header":"h","options":null}]}}}`)) != nil {
		t.Fatal("null options accepted")
	}
	if ParsePermissionMeta(decode(t, `{"other":{}}`)) != nil || ParsePermissionMeta(nil) != nil {
		t.Fatal("non-question meta")
	}
}
